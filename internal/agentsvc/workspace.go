//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/childproc"
	"kong/internal/kongproto"
)

// Workspace is what a chat does with the checkouts of its project. The project
// is a folder of this computer, or of another one that then does the work
// (docs/specs/chat-home.md 4.3). Nothing outside this file asks which it is.
type Workspace interface {
	// Ready returns why no worktree can be made, if so.
	Ready() error
	// Settings returns the worktree settings of the project.
	Settings(ctx context.Context) (agentproto.ResolvedWorktreeSettings, error)
	// Use notes that the chat works in the checkout at path, or in the
	// project's own folder without one, and returns its branch.
	Use(ctx context.Context, path string) (branch string, err error)
	// IsGit reports whether the project is a Git repository.
	IsGit() bool
	// Changed returns the branch of a checkout and up to 50 changed files, as
	// Git lists them.
	Changed(ctx context.Context, path string) (branch string, files []string, err error)
	// Unmerged reports whether a checkout holds work that is merged nowhere:
	// changes that are not committed, or commits no other branch has.
	Unmerged(ctx context.Context, path string) (bool, error)
	// NewWorktree makes a worktree for the chat.
	NewWorktree(ctx context.Context, strategy agentproto.WorkspaceStrategy) (agentproto.CreateWorktreeOutput, error)
	// RenameBranch renames the branch of the chat's worktree and returns the
	// name it got. A name that is taken gets a number, unless exact is set.
	RenameBranch(ctx context.Context, worktree agentproto.CreateWorktreeOutput, to string, exact bool) (string, error)
	// RemoveWorktree removes a worktree that NewWorktree made. The branch goes
	// with it only when it was made with it.
	RemoveWorktree(ctx context.Context, worktree agentproto.CreateWorktreeOutput) error
	// RunSetup starts the project's setup script in a worktree. It returns
	// nothing when the project has none.
	RunSetup(ctx context.Context, path, branch, baseRef string, onLine func(string)) (*WorktreeSetupScriptRun, error)
	// StopSetup closes the terminal of a setup script.
	StopSetup(terminalID string)
}

// workspaceOf returns the workspace of a chat. proj is its project as
// FindSession returns it.
func (s *Service) workspaceOf(sess agentproto.Session, proj agentproto.Project) Workspace {
	if sess.ProjectHost != "" {
		return lentWorkspace{s: s, sess: sess}
	}
	return localWorkspace{s: s, sessionID: sess.ID, proj: proj}
}

// localWorkspace is a project in a folder of this computer. The chat can live
// on another computer.
type localWorkspace struct {
	s         *Service
	sessionID string
	proj      agentproto.Project
}

func (w localWorkspace) Ready() error {
	if w.s.Worktrees() == nil {
		return errors.New("worktree manager is unavailable")
	}
	return nil
}

func (w localWorkspace) Settings(context.Context) (agentproto.ResolvedWorktreeSettings, error) {
	return w.s.ResolveWorktreeSettings(w.proj.ID), nil
}

func (w localWorkspace) Use(ctx context.Context, path string) (string, error) {
	return currentGitBranchQuick(ctx, firstNonEmptyString(path, w.proj.RootPath)), nil
}

func (w localWorkspace) IsGit() bool { return hasLocalGitDirFast(w.proj.RootPath) }

func (w localWorkspace) Changed(ctx context.Context, path string) (string, []string, error) {
	dir := firstNonEmptyString(path, w.proj.RootPath)
	branch := currentGitBranchQuick(ctx, dir)
	cmd := childproc.Command(ctx, "git", "status", "--porcelain", "--untracked-files=normal")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return branch, nil, err
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" && len(files) < 50 {
			files = append(files, line)
		}
	}
	return branch, files, nil
}

func (w localWorkspace) Unmerged(ctx context.Context, path string) (bool, error) {
	return checkoutUnmerged(ctx, path)
}

func (w localWorkspace) NewWorktree(ctx context.Context, strategy agentproto.WorkspaceStrategy) (agentproto.CreateWorktreeOutput, error) {
	if err := w.Ready(); err != nil {
		return agentproto.CreateWorktreeOutput{}, err
	}
	branch := strings.TrimSpace(strategy.Branch)
	existed := gitBranchExistsLocal(w.proj.RootPath, branch)
	lease, err := w.s.Worktrees().Acquire(ctx, WorktreeAcquireOptions{
		ProjectID:         w.proj.ID,
		ProjectRoot:       w.proj.RootPath,
		SessionID:         w.sessionID,
		Origin:            agentproto.WorktreeOriginSession,
		Branch:            branch,
		BaseRef:           strings.TrimSpace(strategy.BaseRef),
		StartFromOrigin:   strategy.StartFromOrigin,
		UseBranchHashPath: true,
	})
	if err != nil {
		return agentproto.CreateWorktreeOutput{}, err
	}
	return agentproto.CreateWorktreeOutput{Path: lease.Path, LeaseID: lease.ID, Branch: lease.Branch, NewBranch: !existed}, nil
}

func (w localWorkspace) RenameBranch(ctx context.Context, worktree agentproto.CreateWorktreeOutput, to string, exact bool) (string, error) {
	renamed, err := w.s.renameWorktreeBranch(ctx, worktree.Path, worktree.Branch, to, exact)
	if err != nil {
		return "", err
	}
	if updater, ok := w.s.Worktrees().(worktreeLeaseBranchUpdater); ok {
		updater.UpdateLeaseBranch(worktree.LeaseID, renamed)
	}
	w.s.syncRenamedBranchAcrossSessions(worktree.Path, worktree.Branch, renamed)
	return renamed, nil
}

func (w localWorkspace) RemoveWorktree(ctx context.Context, worktree agentproto.CreateWorktreeOutput) error {
	err := w.s.ReleaseWorktree(ctx, worktree.LeaseID, true)
	if worktree.NewBranch && worktree.Branch != "" && w.proj.RootPath != "" {
		w.s.deleteBranchBestEffort(w.proj.RootPath, worktree.Branch)
	}
	return err
}

func (w localWorkspace) RunSetup(ctx context.Context, path, branch, baseRef string, onLine func(string)) (*WorktreeSetupScriptRun, error) {
	script, ok := FindWorktreeSetupScript(w.proj.Scripts)
	w.s.wt.worktreeLaunchMu.Lock()
	pty := w.s.wt.worktreeSetupPTY
	w.s.wt.worktreeLaunchMu.Unlock()
	if !ok || pty == nil {
		return nil, nil
	}
	return NewWorktreeSetupScriptRunner(pty).Start(ctx, WorktreeSetupScriptInput{
		SessionID:    w.sessionID,
		ProjectRoot:  w.proj.RootPath,
		WorktreePath: path,
		Branch:       branch,
		BaseRef:      strings.TrimSpace(baseRef),
		Script:       script,
		OnOutputLine: onLine,
	})
}

func (w localWorkspace) StopSetup(terminalID string) {
	w.s.wt.worktreeLaunchMu.Lock()
	pty := w.s.wt.worktreeSetupPTY
	w.s.wt.worktreeLaunchMu.Unlock()
	if pty != nil && terminalID != "" {
		pty.Close(terminalID)
	}
}

// lentWorkspace is a project on another computer, used by a chat of this one.
type lentWorkspace struct {
	s    *Service
	sess agentproto.Session
}

const (
	// lentCheckoutWait is how long the project's computer has for a quick
	// answer about a checkout.
	lentCheckoutWait = 25 * time.Second
	// lentSetupRetry is how long to wait before asking again for the output of
	// a setup script after the other computer did not answer.
	lentSetupRetry = 2 * time.Second
)

func (w lentWorkspace) call(ctx context.Context, in agentproto.CheckoutInput) (agentproto.CheckoutOutput, error) {
	h := w.s.attachedHooks()
	if h.Checkout == nil {
		return agentproto.CheckoutOutput{}, fmt.Errorf("%s: this computer cannot open folders of other computers", kongproto.ErrCodeMountUnavailable)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, lentCheckoutWait)
	defer cancel()
	chat := in.Chat
	in.Chat = w.s.loanRequest(w.sess, w.sess.RuntimeModeFor(""))
	in.Chat.WorktreePath, in.Chat.WorktreeLeaseID = chat.WorktreePath, chat.WorktreeLeaseID
	return h.Checkout(ctx, w.sess.ProjectHost, in)
}

func (w lentWorkspace) Ready() error { return nil }

func (w lentWorkspace) Settings(ctx context.Context) (agentproto.ResolvedWorktreeSettings, error) {
	out, err := w.call(ctx, agentproto.CheckoutInput{Do: agentproto.CheckoutSettings})
	if err != nil {
		return agentproto.ResolvedWorktreeSettings{}, err
	}
	if out.Settings == nil {
		return agentproto.ResolvedWorktreeSettings{}, errors.New("the project's computer did not send its worktree settings")
	}
	return *out.Settings, nil
}

func (w lentWorkspace) Use(ctx context.Context, path string) (string, error) {
	out, err := w.call(ctx, agentproto.CheckoutInput{Do: agentproto.CheckoutUse, Chat: agentproto.AttachWorkspaceInput{WorktreePath: path}})
	return out.Branch, err
}

// lentGit asks for what IsGit knows once the folder is open.
func (w lentWorkspace) lentGit(ctx context.Context) (bool, error) {
	out, err := w.call(ctx, agentproto.CheckoutInput{Do: agentproto.CheckoutUse})
	return out.Git, err
}

func (w lentWorkspace) IsGit() bool {
	return w.sess.AttachedWorkspace != nil && w.sess.AttachedWorkspace.Git
}

func (w lentWorkspace) Changed(ctx context.Context, path string) (string, []string, error) {
	out, err := w.call(ctx, agentproto.CheckoutInput{Do: agentproto.CheckoutStatus, Path: path})
	return out.Branch, out.Changed, err
}

func (w lentWorkspace) Unmerged(ctx context.Context, path string) (bool, error) {
	out, err := w.call(ctx, agentproto.CheckoutInput{Do: agentproto.CheckoutMerged, Path: path})
	return !out.Merged, err
}

func (w lentWorkspace) NewWorktree(ctx context.Context, strategy agentproto.WorkspaceStrategy) (agentproto.CreateWorktreeOutput, error) {
	h := w.s.attachedHooks()
	if h.NewWorktree == nil {
		return agentproto.CreateWorktreeOutput{}, fmt.Errorf("%s: this computer cannot open folders of other computers", kongproto.ErrCodeMountUnavailable)
	}
	out, err := h.NewWorktree(ctx, w.sess.ProjectHost, agentproto.CreateWorktreeInput{
		Chat:            w.s.loanRequest(w.sess, w.sess.RuntimeModeFor("")),
		Branch:          strings.TrimSpace(strategy.Branch),
		BaseRef:         strings.TrimSpace(strategy.BaseRef),
		StartFromOrigin: strategy.StartFromOrigin,
	})
	if err != nil {
		// The other computer may have finished while the answer was lost or
		// nobody waited for it any more.
		go func() { _ = w.RemoveWorktree(context.WithoutCancel(ctx), agentproto.CreateWorktreeOutput{}) }()
	}
	return out, err
}

func (w lentWorkspace) RenameBranch(ctx context.Context, worktree agentproto.CreateWorktreeOutput, to string, exact bool) (string, error) {
	out, err := w.call(ctx, agentproto.CheckoutInput{
		Do: agentproto.CheckoutRename, Path: worktree.Path, LeaseID: worktree.LeaseID, Branch: worktree.Branch, NewBranch: to, ExactName: exact,
	})
	if err != nil {
		return "", err
	}
	_, _, err = w.s.UpdateSessionWorkspace(w.sess.ID, agentproto.SessionWorkspacePatch{Branch: &out.Branch, ExpectedWorktreePath: &worktree.Path})
	return out.Branch, err
}

func (w lentWorkspace) RemoveWorktree(ctx context.Context, worktree agentproto.CreateWorktreeOutput) error {
	in := agentproto.CheckoutInput{Do: agentproto.CheckoutRemove, LeaseID: worktree.LeaseID}
	if worktree.NewBranch {
		in.Branch = worktree.Branch
	}
	_, err := w.call(ctx, in)
	return err
}

func (w lentWorkspace) RunSetup(ctx context.Context, path, branch, baseRef string, onLine func(string)) (*WorktreeSetupScriptRun, error) {
	started := time.Now()
	out, err := w.call(ctx, agentproto.CheckoutInput{Do: agentproto.CheckoutSetupStart, Path: path, Branch: branch, BaseRef: baseRef})
	if err != nil || out.Setup == nil {
		return nil, err
	}
	done := make(chan WorktreeSetupScriptCompletion, 1)
	go func() {
		defer close(done)
		done <- WorktreeSetupScriptCompletion{ExitCode: w.followSetup(ctx, out.Setup.TerminalID, onLine), Duration: time.Since(started)}
	}()
	return &WorktreeSetupScriptRun{
		TerminalID: out.Setup.TerminalID,
		ScriptName: out.Setup.Name,
		Command:    out.Setup.Command,
		Async:      out.Setup.Async,
		Done:       done,
	}, nil
}

// followSetup passes the output of a setup script on until it is over, and
// returns its exit code. A connection that breaks is waited for as long as the
// other computer would lend a folder.
func (w lentWorkspace) followSetup(ctx context.Context, terminalID string, onLine func(string)) *int {
	after, heard := 0, time.Now()
	for ctx.Err() == nil && !w.s.isClosed() {
		out, err := w.call(ctx, agentproto.CheckoutInput{Do: agentproto.CheckoutSetupRead, TerminalID: terminalID, After: after})
		if err != nil {
			var answer *kongproto.APIError
			if errors.As(err, &answer) && answer.Code == kongproto.ErrCodeNotFound || time.Since(heard) > lentHeardFor {
				return nil
			}
			select {
			case <-ctx.Done():
			case <-time.After(lentSetupRetry):
			}
			continue
		}
		after, heard = out.Next, time.Now()
		for _, line := range out.Lines {
			if onLine != nil {
				onLine(line)
			}
		}
		if out.Done {
			return out.ExitCode
		}
	}
	return nil
}

func (w lentWorkspace) StopSetup(terminalID string) {
	if terminalID != "" {
		_, _ = w.call(context.Background(), agentproto.CheckoutInput{Do: agentproto.CheckoutSetupStop, TerminalID: terminalID})
	}
}
