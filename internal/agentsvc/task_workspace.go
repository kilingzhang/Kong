//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
)

func automaticTaskSelection(opts agentproto.CreateSessionOptions) bool {
	if opts.UserSelection != nil && strings.TrimSpace(opts.UserSelection.ServerID) != "" {
		return false
	}
	return opts.DeviceRequirements != nil || (opts.UserSelection != nil && opts.UserSelection.DeviceRequirements != nil)
}

func (s *Service) prepareTaskWorktree(ctx context.Context, opts agentproto.CreateSessionOptions, strategy agentproto.WorkspaceStrategy) (agentproto.CreateSessionOptions, *WorktreeLease, error) {
	project, ok := s.store.FindProject(opts.ProjectID)
	if !ok {
		return opts, nil, ErrProjectNotFound
	}
	manager := s.Worktrees()
	if manager == nil {
		return opts, nil, errors.New("worktree manager is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lease, err := manager.Acquire(ctx, WorktreeAcquireOptions{
		ProjectID: project.ID, ProjectRoot: project.RootPath,
		Branch: strings.TrimSpace(strategy.Branch), BaseRef: strings.TrimSpace(strategy.BaseRef),
		StartFromOrigin: strategy.StartFromOrigin, Origin: agentproto.WorktreeOriginSession,
	})
	if err != nil {
		return opts, nil, fmt.Errorf("prepare task workspace: %w", err)
	}
	opts.WorktreeLeaseID = lease.ID
	opts.WorktreePath = lease.Path
	if strings.TrimSpace(lease.ID) == "" || strings.TrimSpace(lease.Path) == "" {
		_ = s.ReleaseWorktree(ctx, lease.ID, true)
		return opts, nil, errors.New("worktree manager returned an unprepared workspace")
	}
	selected, err := s.selectSessionDevice(ctx, opts, project)
	if err == nil {
		_, hasScript := FindWorktreeSetupScript(project.Scripts)
		if hasScript && selected.UserSelection != nil && selected.UserSelection.ServerID != "local" {
			err = errors.New("automatic remote worktree execution requires a workspace already prepared on the selected device")
		} else if hasScript {
			s.wt.worktreeLaunchMu.Lock()
			setupUnavailable := s.wt.worktreeSetupPTY == nil
			s.wt.worktreeLaunchMu.Unlock()
			if setupUnavailable {
				err = errors.New("task worktree setup requires a terminal service")
			}
		}
	}
	if err != nil {
		_ = s.ReleaseWorktree(ctx, lease.ID, true)
		return opts, nil, err
	}
	return selected, &lease, nil
}
