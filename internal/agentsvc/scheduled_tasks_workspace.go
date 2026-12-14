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

func (s *Service) createScheduledTaskSession(ctx context.Context, task agentproto.ScheduledTask, project agentproto.Project) (agentproto.Session, error) {
	opts := agentproto.CreateSessionOptions{
		DeviceRequirements: task.DeviceRequirements, UserSelection: task.UserSelection,
		ProjectID: project.ID, Title: task.Title, Engine: task.Engine, Model: task.Model,
		ReasoningEffort: task.ReasoningEffort, ServiceTier: task.ServiceTier,
		RuntimeMode: task.RuntimeMode, ScheduledTaskID: task.ID,
	}
	s.botRoutineSessionOptions(task, &opts)
	workspace := agentproto.NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy)
	if automaticTaskSelection(opts) {
		strategy := agentproto.WorkspaceStrategy{Type: agentproto.WorkspaceStrategyLocal}
		switch workspace.Type {
		case agentproto.ScheduledWorkspaceWorktree:
			if !s.isNonGitOrSystemProject(project.ID) {
				strategy.Type = agentproto.WorkspaceStrategyWorktree
				strategy.BaseRef = workspace.BaseRef
				strategy.StartFromOrigin = workspace.StartFromOrigin
			}
		case agentproto.ScheduledWorkspaceExistingWorktree:
			strategy.Type = agentproto.WorkspaceStrategyExistingWorktree
			strategy.WorktreePath = workspace.WorktreePath
		}
		session, _, err := s.LaunchSessionWithWorkspace(ctx, agentproto.LaunchSessionWithWorkspaceOptions{Create: opts, Strategy: strategy})
		return session, err
	}
	switch workspace.Type {
	case agentproto.ScheduledWorkspaceExistingWorktree:
		if strings.TrimSpace(workspace.WorktreePath) == "" {
			return agentproto.Session{}, errors.New("checkout path is required")
		}
		if info, err := os.Stat(workspace.WorktreePath); err != nil {
			return agentproto.Session{}, fmt.Errorf("checkout path unavailable: %w", err)
		} else if !info.IsDir() {
			return agentproto.Session{}, errors.New("checkout path is not a directory")
		}
		opts.WorktreePath = workspace.WorktreePath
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
