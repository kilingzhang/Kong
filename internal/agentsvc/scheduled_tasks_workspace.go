//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"strings"
)

// createScheduledTaskSession makes the chat of a run. Its project may be on
// another computer, which then makes the worktree.
func (s *Service) createScheduledTaskSession(ctx context.Context, task agentproto.ScheduledTask) (agentproto.Session, error) {
	opts := agentproto.CreateSessionOptions{
		UserSelection: task.UserSelection,
		ProjectID:     task.ProjectID, ProjectHost: task.ProjectHost, Title: task.Title, Engine: task.Engine, Model: task.Model,
		ReasoningEffort: task.ReasoningEffort, ServiceTier: task.ServiceTier,
		RuntimeMode: task.RuntimeMode, ScheduledTaskID: task.ID, Issue: issueOfRun(task),
	}
	workspace := agentproto.NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy)
	if workspace.Type == agentproto.ScheduledWorkspaceExistingWorktree {
		opts.WorktreePath = strings.TrimSpace(workspace.WorktreePath)
		if opts.WorktreePath == "" {
			return agentproto.Session{}, errors.New("checkout path is required")
		}
	}
	if task.ProjectHost != "" {
		return s.createLentTaskSession(ctx, opts, workspace)
	}
	project, ok := s.store.FindProject(task.ProjectID)
	if !ok {
		return agentproto.Session{}, ErrProjectNotFound
	}
	switch workspace.Type {
	case agentproto.ScheduledWorkspaceExistingWorktree:
		if info, err := os.Stat(opts.WorktreePath); err != nil {
			return agentproto.Session{}, fmt.Errorf("checkout path unavailable: %w", err)
		} else if !info.IsDir() {
			return agentproto.Session{}, errors.New("checkout path is not a directory")
		}
	case agentproto.ScheduledWorkspaceWorktree:
		if manager := s.Worktrees(); manager != nil && !s.isNonGitOrSystemProject(project.ID) {
			lease, err := manager.Acquire(ctx, WorktreeAcquireOptions{
				ProjectID: project.ID, ProjectRoot: project.RootPath, BaseRef: strings.TrimSpace(workspace.BaseRef),
				StartFromOrigin: workspace.StartFromOrigin, MemberName: "sched",
			})
			if err == nil {
				opts.WorktreeLeaseID = lease.ID
				opts.WorktreePath = lease.Path
			}
		}
	}
	session, _, err := s.CreateSessionWithContext(ctx, opts)
	if err != nil && opts.WorktreeLeaseID != "" {
		_ = s.ReleaseWorktree(ctx, opts.WorktreeLeaseID, true)
	}
	return session, err
}

func (s *Service) createLentTaskSession(ctx context.Context, opts agentproto.CreateSessionOptions, workspace agentproto.ScheduledTaskWorkspaceStrategy) (agentproto.Session, error) {
	sess, _, err := s.CreateSessionWithContext(ctx, opts)
	if err != nil || workspace.Type != agentproto.ScheduledWorkspaceWorktree {
		return sess, err
	}
	lent := lentWorkspace{s: s, sess: sess}
	git, err := lent.lentGit(ctx)
	if err == nil && !git {
		return sess, nil
	}
	var settings agentproto.ResolvedWorktreeSettings
	if err == nil {
		settings, err = lent.Settings(ctx)
	}
	if err == nil {
		var made agentproto.CreateWorktreeOutput
		made, err = lent.NewWorktree(ctx, agentproto.WorkspaceStrategy{
			Branch:  BuildTemporaryWorktreeBranchName(settings.BranchNamingMode, settings.BranchNamePrefix),
			BaseRef: workspace.BaseRef, StartFromOrigin: workspace.StartFromOrigin,
		})
		if err == nil {
			sess, _, err = s.UpdateSessionWorkspace(sess.ID, agentproto.SessionWorkspacePatch{WorktreePath: &made.Path, WorktreeLeaseID: &made.LeaseID, Branch: &made.Branch})
		}
	}
	if err != nil {
		// Without its worktree the run would change the user's own checkout.
		_, _ = s.DeleteSession(context.WithoutCancel(ctx), sess.ID)
		return agentproto.Session{}, fmt.Errorf("no worktree for this run: %w", err)
	}
	return sess, nil
}
