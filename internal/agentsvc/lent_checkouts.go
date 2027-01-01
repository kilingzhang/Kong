//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// This is what the computer that holds a project does with its checkouts for
// chats that live on other computers (docs/specs/chat-home.md 4.3). It answers
// the calls of lentWorkspace with a localWorkspace.

const (
	// lentSetupReadWait is how long a read of a setup script's output waits
	// for more of it.
	lentSetupReadWait = 10 * time.Second
	// lentSetupKept is how many lines of output are kept for the next read,
	// and lentSetupLife how long a finished run can still be read.
	lentSetupKept = 2000
	lentSetupLife = 10 * time.Minute
)

// lentSetup is a setup script that runs here for a chat on another computer.
type lentSetup struct {
	sessionID string
	stop      context.CancelFunc

	mu      sync.Mutex
	lines   []string
	dropped int
	done    bool
	code    *int
	news    chan struct{}
}

func (l *lentSetup) change(fn func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn()
	close(l.news)
	l.news = make(chan struct{})
}

func (l *lentSetup) add(line string) {
	l.change(func() {
		l.lines = append(l.lines, line)
		if over := len(l.lines) - lentSetupKept; over > 0 {
			l.lines, l.dropped = l.lines[over:], l.dropped+over
		}
	})
}

// read returns the lines after the first after ones, and waits for some when
// there are none yet.
func (l *lentSetup) read(ctx context.Context, after int) agentproto.CheckoutOutput {
	wait := time.NewTimer(lentSetupReadWait)
	defer wait.Stop()
	for {
		l.mu.Lock()
		from, end, news := max(after-l.dropped, 0), l.dropped+len(l.lines), l.news
		out := agentproto.CheckoutOutput{Next: max(after, end), Done: l.done, ExitCode: l.code}
		if from < len(l.lines) {
			out.Lines = append(out.Lines, l.lines[from:]...)
		}
		l.mu.Unlock()
		if len(out.Lines) > 0 || out.Done {
			return out
		}
		select {
		case <-news:
		case <-wait.C:
			return out
		case <-ctx.Done():
			return out
		}
	}
}

func (s *Service) lentSetup(terminalID string) *lentSetup {
	s.wt.worktreeLaunchMu.Lock()
	defer s.wt.worktreeLaunchMu.Unlock()
	return s.wt.lentSetups[terminalID]
}

func (s *Service) forgetLentSetup(terminalID string) {
	s.wt.worktreeLaunchMu.Lock()
	defer s.wt.worktreeLaunchMu.Unlock()
	delete(s.wt.lentSetups, terminalID)
}

// lentTo returns the project here that a chat of another computer works on.
func (s *Service) lentTo(chat agentproto.AttachWorkspaceInput) (localWorkspace, error) {
	proj, ok := s.store.FindProject(strings.TrimSpace(chat.ProjectID))
	if !ok {
		return localWorkspace{}, ErrProjectNotFound
	}
	if loan, ok := s.store.Loan(chat.SessionID); ok && (loan.ChatHost != chat.ChatHost || loan.ProjectID != proj.ID) {
		return localWorkspace{}, ErrSessionNotFound
	}
	return localWorkspace{s: s, sessionID: strings.TrimSpace(chat.SessionID), proj: proj}, nil
}

// NewWorktreeFor makes a worktree here for a chat on another computer.
func (s *Service) NewWorktreeFor(ctx context.Context, in agentproto.CreateWorktreeInput) (agentproto.CreateWorktreeOutput, error) {
	w, err := s.lentTo(in.Chat)
	if err != nil {
		return agentproto.CreateWorktreeOutput{}, err
	}
	in.Chat.WorktreePath, in.Chat.WorktreeLeaseID = "", ""
	if _, err := s.LendWorkspace(ctx, in.Chat); err != nil {
		return agentproto.CreateWorktreeOutput{}, err
	}
	made, err := w.NewWorktree(ctx, agentproto.WorkspaceStrategy{Branch: in.Branch, BaseRef: in.BaseRef, StartFromOrigin: in.StartFromOrigin})
	if err != nil {
		return made, err
	}
	if err = ctx.Err(); err == nil {
		_, err = s.moveLoan(in.Chat.SessionID, agentproto.SessionWorkspacePatch{WorktreePath: &made.Path, WorktreeLeaseID: &made.LeaseID, Branch: &made.Branch})
	}
	if err != nil {
		_ = w.RemoveWorktree(context.WithoutCancel(ctx), made)
		return agentproto.CreateWorktreeOutput{}, err
	}
	s.recordLentFilesEarly(w.sessionID)
	return made, nil
}

// CheckoutFor does something with a checkout here for a chat on another
// computer.
func (s *Service) CheckoutFor(ctx context.Context, in agentproto.CheckoutInput) (out agentproto.CheckoutOutput, err error) {
	w, err := s.lentTo(in.Chat)
	if err != nil {
		return out, err
	}
	switch in.Do {
	case agentproto.CheckoutSettings:
		settings, err := w.Settings(ctx)
		return agentproto.CheckoutOutput{Settings: &settings}, err

	case agentproto.CheckoutUse:
		lent, err := s.LendWorkspace(ctx, in.Chat)
		return agentproto.CheckoutOutput{Branch: lent.Branch, Git: lent.Git}, err

	case agentproto.CheckoutStatus:
		out.Branch, out.Changed, err = w.Changed(ctx, in.Path)
		return out, err

	case agentproto.CheckoutMerged:
		unmerged, err := w.Unmerged(ctx, in.Path)
		return agentproto.CheckoutOutput{Merged: err == nil && !unmerged}, err

	case agentproto.CheckoutRename:
		loan, ok := s.store.Loan(w.sessionID)
		if !ok || loan.WorktreePath == "" || normalizeWorktreePathKey(loan.WorktreePath) != normalizeWorktreePathKey(in.Path) {
			return out, ErrWorkspaceConflict
		}
		out.Branch, err = w.RenameBranch(ctx, agentproto.CreateWorktreeOutput{Path: loan.WorktreePath, LeaseID: loan.WorktreeLeaseID, Branch: in.Branch}, in.NewBranch, in.ExactName)
		if err == nil {
			_, err = s.moveLoan(w.sessionID, agentproto.SessionWorkspacePatch{Branch: &out.Branch})
		}
		return out, err

	case agentproto.CheckoutRemove:
		// Only the worktree that was made for this chat, whatever the call
		// says.
		loan, ok := s.store.Loan(w.sessionID)
		if !ok || loan.WorktreeLeaseID == "" || in.LeaseID != "" && in.LeaseID != loan.WorktreeLeaseID {
			return out, nil
		}
		s.stopLentRecord(w.sessionID)
		if err := w.RemoveWorktree(ctx, agentproto.CreateWorktreeOutput{LeaseID: loan.WorktreeLeaseID, Branch: in.Branch, NewBranch: in.Branch != ""}); err != nil {
			return out, err
		}
		none := ""
		_, err = s.moveLoan(w.sessionID, agentproto.SessionWorkspacePatch{WorktreePath: &none, WorktreeLeaseID: &none, Branch: &none})
		return out, err

	case agentproto.CheckoutSetupStart:
		return s.startLentSetup(w, in)

	case agentproto.CheckoutSetupRead, agentproto.CheckoutSetupStop:
		run := s.lentSetup(in.TerminalID)
		if run == nil || run.sessionID != w.sessionID {
			return out, fmt.Errorf("%w: the setup script does not run any more", agentproto.ErrItemNotFound)
		}
		if in.Do == agentproto.CheckoutSetupRead {
			return run.read(ctx, in.After), nil
		}
		run.stop()
		w.StopSetup(in.TerminalID)
		s.forgetLentSetup(in.TerminalID)
		return out, nil
	}
	return out, fmt.Errorf("unknown checkout action %q", in.Do)
}

// startLentSetup runs the setup script of the project. The run outlives the
// call, and its output is read with the calls that follow.
func (s *Service) startLentSetup(w localWorkspace, in agentproto.CheckoutInput) (agentproto.CheckoutOutput, error) {
	ctx, stop := context.WithCancel(s.serviceRunCtx())
	run := &lentSetup{sessionID: w.sessionID, stop: stop, news: make(chan struct{})}
	started, err := w.RunSetup(ctx, in.Path, in.Branch, in.BaseRef, run.add)
	if err != nil || started == nil {
		stop()
		return agentproto.CheckoutOutput{}, err
	}
	s.wt.worktreeLaunchMu.Lock()
	if s.wt.lentSetups == nil {
		s.wt.lentSetups = map[string]*lentSetup{}
	}
	s.wt.lentSetups[started.TerminalID] = run
	s.wt.worktreeLaunchMu.Unlock()
	go func() {
		defer stop()
		end := <-started.Done
		run.change(func() { run.done, run.code = true, end.ExitCode })
		time.AfterFunc(lentSetupLife, func() { s.forgetLentSetup(started.TerminalID) })
	}()
	return agentproto.CheckoutOutput{Setup: &agentproto.WorktreeSetupScriptMeta{
		Name: started.ScriptName, Command: started.Command, TerminalID: started.TerminalID, Async: started.Async,
	}}, nil
}
